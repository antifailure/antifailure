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
import { looksMinted } from './observe.ts';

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

/** PromptGuard knows what a run must not tell a model. */
export class PromptGuard {
  readonly #forms = new Set<string>();
  #pattern: RegExp | undefined;

  /** learn adds values to keep back. A sign in mints some while the run is
   *  going, so this may be called at any time. */
  learn(values: readonly (string | undefined)[]): void {
    for (const value of values) {
      if (typeof value !== 'string') continue;
      for (const form of [value, value.trim(), encodeURIComponent(wellFormed(value))]) {
        if (form.length >= MIN_LENGTH && !ORDINARY.has(form.toLowerCase())) this.#forms.add(form);
      }
    }
    this.#pattern = undefined;
  }

  /** wrap returns a complete that hides before it asks and restores after. */
  wrap(complete: Complete): Complete {
    return async (prompt, config) => {
      const { text, hidden } = this.hide(prompt);
      const answer = answerOf(await complete(text, config));
      return { ...answer, text: restore(answer.text, hidden) };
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
    const pattern = this.#known();
    if (pattern) {
      const parts = text.split(CUT);
      text = parts.map((part, i) => {
        const half = i % 2 === 0 && parts[i + 1] !== undefined ? this.#cutValue(part) : '';
        return half === '' ? part : part.slice(0, -half.length) + mark(half);
      }).join('');
      text = text.replace(pattern, mark);
    }
    text = text.replace(PARAMETER, (_, name: string, value: string) => name + mark(value));
    text = text.replace(ADDRESS, (_, scheme: string, host: string, rest: string) => {
      const at = host.lastIndexOf('@');
      const where = at < 0 ? host : `${mark(host.slice(0, at))}${host.slice(at)}`;
      return scheme + where + rest.split(/([/?&#=])/).map((p) => (looksMinted(p) ? mark(p) : p)).join('');
    });
    return { text, hidden };
  }

  #known(): RegExp | undefined {
    if (this.#forms.size === 0) return undefined;
    // Longest first, so a value that holds another goes as a whole.
    return this.#pattern ??= new RegExp([...this.#forms].sort((a, b) => b.length - a.length)
      .map((f) => f.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('|'), 'gi');
  }

  /** cutValue is the longest start of a known value that a text ends with. */
  #cutValue(text: string): string {
    const end = text.slice(-2_000).toLowerCase();
    let longest = 0;
    for (const form of this.#forms) {
      const low = form.toLowerCase();
      for (let n = Math.min(low.length - 1, end.length); n >= MIN_LENGTH && n > longest; n--) {
        if (end.endsWith(low.slice(0, n))) longest = n;
      }
    }
    return longest === 0 ? '' : text.slice(-longest);
  }
}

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
