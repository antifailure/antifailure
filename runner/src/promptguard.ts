// What a model may be sent. One place, around the one function that sends it.
//
// A page can show the password a run signed in with, in its text, its title, a
// button's name or its own address, and every step of a run sends the page to
// the model. Taking the values out where a prompt is written would need every
// prompt to remember it, so they are taken out where a prompt leaves.
//
// Each value becomes a mark such as [hidden-1]. When the model names a control by
// its mark the name is turned back, so it can still press "Copy key abc123"
// without ever being told the key. The
// cassette sits inside the guard and never sees a value either.

import { answerOf, type Complete } from './model.ts';
import { containsSecret, looksMinted } from './observe.ts';
import { SECRET_SHAPES } from './secretshapes.gen.ts';

/** Shorter values are words and numbers a page is full of. */
const MIN_LENGTH = 4;

/** Values a browser's storage holds by the dozen and that hide nothing. */
const ORDINARY = new Set(['true', 'false', 'null', 'undefined']);

/** What a prompt ends a cut text with, see clip in model.ts. A value cut in two
 *  there is still most of a password. */
const CUT = /(\n\.\.\. \(\d+ more characters\))/;

/** A parameter of an address, in a query or in a fragment. */
const PARAMETER = /([?&#;][^\s=&"'<>#?]{1,80}=)([^\s&"'<>#]+)/g;
const ADDRESS = /\b(https?:\/\/)([^\s"'<>/?#]+)([^\s"'<>]*)/gi;

/** A word of a page. One with an escape in it, or with a plus, which is a space
 *  in a form, can hold a value written in more ways than can be listed. */
const WORD = /[^\s"'<>]+/g;

/** The shapes the engine takes out of its own output, from its one list. */
const SHAPES = SECRET_SHAPES.map((s) => ({ pattern: new RegExp(s.source, `g${s.flags}`), group: s.group }));

/** A private key, also one whose end was cut off, which the shapes know only the
 *  first line of. */
const KEY_BLOCK = /-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----(?:\s*[A-Za-z0-9+/=]{16,})*(?:\s*-----END [A-Z0-9 ]*PRIVATE KEY-----)?/g;

/** PromptGuard knows what a run must not tell a model. */
export class PromptGuard {
  readonly #values = new Set<string>();
  #pattern: RegExp | undefined;

  /** learn adds values to keep back. A sign in mints some while the run is
   *  going, so this may be called at any time. */
  learn(values: readonly (string | undefined)[]): void {
    for (const value of values) {
      const own = wellFormed(value ?? '').trim();
      if (own.length >= MIN_LENGTH && !ORDINARY.has(own.toLowerCase())) this.#values.add(own);
    }
    this.#pattern = undefined;
  }

  /** wrap returns a complete that hides before it asks and restores after. */
  wrap(complete: Complete): Complete {
    return async (prompt, config) => {
      const { text, hidden } = this.hide(prompt);
      const answer = answerOf(await complete(text, config));
      if (hidden.length === 0) return answer;
      return { ...answer, text: restore(answer.text, hidden), marked: answer.text };
    };
  }

  /** hide takes the known values out of a text, and the values out of every
   *  address in it. Parameter names stay, because a page is often told apart by
   *  them and they are not secret. */
  hide(prompt: string): { readonly text: string; readonly hidden: readonly string[] } {
    const hidden: string[] = [];
    const mark = (value: string): string => {
      const at = hidden.indexOf(value);
      return `[hidden-${at >= 0 ? at + 1 : hidden.push(value)}]`;
    };
    let text = prompt;
    const known = [...this.#values];
    const pattern = this.#known();
    if (pattern) {
      const parts = text.split(CUT);
      text = parts.map((part, i) => {
        const half = i % 2 === 0 && parts[i + 1] !== undefined ? this.#cutValue(part) : '';
        return half === '' ? part : part.slice(0, -half.length) + mark(half);
      }).join('');
      // Escaped text first, piece by piece, so that a value is hidden whole and
      // not only the part of it that was not escaped.
      text = text.replace(WORD, (token) => {
        if (!/[%+]/.test(token) || !containsSecret(token, known)) return token;
        const pieces = token.split(/([/?&#=;,:])/).map((p) => (containsSecret(p, known) ? mark(p) : p)).join('');
        return containsSecret(pieces, known) ? mark(token) : pieces;
      });
      text = text.replace(pattern, (value) => mark(value));
    }
    text = text.replace(KEY_BLOCK, (key) => mark(key));
    for (const { pattern: shape, group } of SHAPES) {
      text = text.replace(shape, (...found: unknown[]) => {
        const whole = found[0] as string;
        if (group === 0) return mark(whole);
        const value = found[group] as string;
        const at = whole.lastIndexOf(value);
        return MARK.test(value) ? whole : whole.slice(0, at) + mark(value) + whole.slice(at + value.length);
      });
    }
    text = text.replace(PARAMETER, (_, name: string, value: string) => name + (MARK.test(value) ? value : mark(value)));
    text = text.replace(ADDRESS, (_, scheme: string, host: string, rest: string) => {
      const at = host.lastIndexOf('@');
      const where = at < 0 ? host : `${mark(host.slice(0, at))}${host.slice(at)}`;
      return scheme + where + rest.split(/([/?&#=])/).map((p) => (looksMinted(p) ? mark(p) : p)).join('');
    });
    return { text, hidden };
  }

  #known(): RegExp | undefined {
    if (this.#values.size === 0) return undefined;
    // Longest first, so a value that holds another goes as a whole. A seed or a
    // code is often shown in groups: "JBSW Y3DP", "482 913".
    return this.#pattern ??= new RegExp([...this.#values].sort((a, b) => b.length - a.length)
      .map((v) => (/^[A-Za-z0-9]{6,}$/.test(v)
        ? [...v].join('[ -]?') : v.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'))).join('|'), 'gi');
  }

  /** cutValue is the longest start of a known value that a text ends with. */
  #cutValue(text: string): string {
    const end = text.slice(-2_000).toLowerCase();
    let longest = 0;
    for (const form of this.#values) {
      const low = form.toLowerCase();
      for (let n = Math.min(low.length - 1, end.length); n >= MIN_LENGTH && n > longest; n--) {
        if (end.endsWith(low.slice(0, n))) longest = n;
      }
    }
    return longest === 0 ? '' : text.slice(-longest);
  }
}

/** A value that is nothing but a mark already. */
const MARK = /^\[hidden-\d+\]$/;

/** restore puts the values back into the NAME a model asked for, so it is the
 *  name on the page again. What it asks to type stays a mark, because a comment
 *  on the page could otherwise have the password typed into a field, and so does
 *  its reason, because that is written down. */
function restore(answer: string, hidden: readonly string[]): string {
  return answer.replace(/"target"\s*:\s*"(?:[^"\\]|\\.)*"/g, (target) =>
    // Last first, because a later value can hold the mark of an earlier one.
    hidden.reduceRight((text, value, n) =>
      text.replaceAll(`[hidden-${n + 1}]`, () => JSON.stringify(value).slice(1, -1)), target));
}

/** wellFormed replaces half of a character, which cannot be encoded. */
function wellFormed(text: string): string {
  return text.replace(/[\uD800-\uDFFF]/gu, '\uFFFD');
}
