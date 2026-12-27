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
const CUT = /(\n(?:\.\.\. \(\d+ more characters\)|\[\d+ characters left out here\]\n))/;

/** A parameter of an address, in a query or in a fragment. */
const PARAMETER = /([?&#;][^\s=&"'<>#?]{1,80}=)([^\s&"'<>#]+)/g;
const ADDRESS = /\b(https?:\/\/)([^\s"'<>/?#]+)([^\s"'<>]*)/gi;

/** What a sentence goes on with after a value: "Shorten https://x.test/?from=mail." */
const CLOSING = /[.,:;!?)]+$/;

/** Where somebody types something secret, and where an address that holds one. */
const SECRET_FIELD = /pass|secret|token|credential|signature|\b(?:key|pin|code)\b/i;
const ADDRESS_FIELD = /\bur[il]\b|address|link|connection|\bdsn\b|database|endpoint|webhook|feed|repo|source|remote|host|server/i;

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
    const guarded: Complete = async (prompt, config) => {
      const task = config.task ?? '';
      this.learn(namedIn(task));
      const { text, hidden, secret } = this.hide(wellFormed(prompt));
      const answer = answerOf(await complete(text, config));
      if (hidden.length === 0) return answer;
      return { ...answer, text: restore(answer.text, hidden, secret, task, prompt), marked: answer.text, clean: (line) => this.hide(line).text };
    };
    guarded.typed = (value) => {
      // Unlike incidental browser storage, any input can be a secret.
      const input = wellFormed(value);
      for (const part of [input, ...input.split(/\r?\n/)]) {
        const trimmed = part.trim();
        if (trimmed) this.#values.add(trimmed);
      }
      this.#pattern = undefined;
    };
    return guarded;
  }

  /** hide takes the known values out of a text, and the values out of every
   *  address in it. Parameter names stay, because a page is often told apart by
   *  them and they are not secret. */
  hide(prompt: string): { readonly text: string; readonly hidden: readonly string[]; readonly secret: ReadonlySet<string> } {
    const hidden: string[] = []; const secret = new Set<string>();
    const mark = (value: string): string => {
      const at = hidden.indexOf(value);
      return `[hidden-${at >= 0 ? at + 1 : hidden.push(value)}]`;
    };
    const key = (value: string): string => { secret.add(value); return mark(value); };
    // The full stop after an address is the sentence's and not the address's.
    const seal = (part: string, as: (value: string) => string): string => {
      const value = part.replace(CLOSING, '');
      return value === '' || MARK.test(value) ? part : as(value) + part.slice(value.length);
    };
    // The numbers are for this prompt. One from an earlier step, in what was done
    // so far or written on the page, would stand for another value now.
    let text = prompt.replace(/\[hidden-\d+\]/g, '[hidden]');
    const known = [...this.#values];
    const pattern = this.#known();
    if (pattern) {
      const parts = text.split(CUT);
      text = parts.map((part, i) => {
        if (i % 2) return part;
        const left = parts[i - 1]?.endsWith(']\n') ? this.#cutValue(part, true) : '';
        const right = parts[i + 1] ? this.#cutValue(part, false) : '';
        return (left ? key(left) : '') + part.slice(left.length, part.length - right.length) + (right ? key(right) : '');
      }).join('');
      // Escaped text first, piece by piece, so that a value is hidden whole and
      // not only the part of it that was not escaped.
      text = text.replace(WORD, (token) => {
        if (!/[%+]/.test(token) || !containsSecret(token, known)) return token;
        const pieces = token.split(/([/?&#=;,:])/).map((p) => (containsSecret(p, known) ? key(p) : p)).join('');
        return containsSecret(pieces, known) ? key(token) : pieces;
      });
      text = text.replace(pattern, (value) => key(value));
    }
    text = text.replace(KEY_BLOCK, (block) => key(block));
    for (const { pattern: shape, group } of SHAPES) {
      text = text.replace(shape, (...found: unknown[]) => {
        const whole = found[0] as string;
        if (group === 0) return key(whole);
        const value = found[group] as string;
        const at = whole.lastIndexOf(value);
        return whole.slice(0, at) + seal(value, key) + whole.slice(at + value.length);
      });
    }
    text = text.replace(PARAMETER, (_, name: string, value: string) => name + seal(value, mark));
    text = text.replace(ADDRESS, (_, scheme: string, host: string, rest: string) => {
      const at = host.lastIndexOf('@');
      const where = at < 0 ? host : `${key(host.slice(0, at))}${host.slice(at)}`;
      return scheme + where + rest.split(/([/?&#=])/).map((p) => (looksMinted(p) ? seal(p, mark) : p)).join('');
    });
    return { text, hidden, secret };
  }

  #known(): RegExp | undefined {
    if (this.#values.size === 0) return undefined;
    // Longest first, so a value that holds another goes as a whole. A seed or a
    // code is often shown in groups: "JBSW Y3DP", "482 913".
    return this.#pattern ??= new RegExp([...this.#values].sort((a, b) => b.length - a.length)
      .map((v) => {
        if (/^[A-Za-z0-9]{6,}$/.test(v)) return [...v].join('(?:\\s+|-)?');
        // A narrow screen can break a value anywhere, not only at a space.
        const wrapped = v.length >= MIN_LENGTH && v.length <= 200 ? '\\s*' : '';
        const literal = v.split(/\s+/).map((part) => [...part].map((c) => c.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join(wrapped)).join('\\s+');
        // A short input such as "a" must not replace letters inside words.
        return v.length < MIN_LENGTH ? '(?<![\\p{L}\\p{N}_])' + literal + '(?![\\p{L}\\p{N}_])' : literal;
      }).join('|'), 'giu');
  }

  /** Hide either edge of a value split by a planner or reader excerpt. */
  #cutValue(text: string, tail: boolean): string {
    // Work in units of one character or one whitespace run, then return
    // the original span so the replacement covers every character.
    const units = text.match(/\s+|\S/g) ?? [];
    const normalized = text.replace(/\s+/g, ' ').toLowerCase();
    let longest = 0;
    for (const form of this.#values) {
      const low = form.replace(/\s+/g, ' ').toLowerCase();
      for (let n = Math.min(normalized.length, low.length); n > longest; n--) {
        if (tail ? normalized.startsWith(low.slice(-n)) : normalized.endsWith(low.slice(0, n))) {
          longest = n;
          break;
        }
      }
    }
    return (tail ? units.slice(0, longest) : units.slice(units.length - longest)).join('');
  }
}

/** A value that is nothing but a mark already. */
const MARK = /^\[hidden(?:-\d+)?\]$/;

/** namedIn is the passwords and keys a task names. A page may print one after it was
 *  typed, there without the word that gives it away here. After "password:" often
 *  comes an ordinary word, and a page is full of those. */
function namedIn(task: string): string[] {
  return SHAPES.filter((s) => s.group > 0).flatMap(({ pattern, group }) => [...task.matchAll(pattern)].map((m) => ({ all: m[0], value: (m[group] ?? '').replace(CLOSING, '') })))
    .filter(({ all, value }) => all.includes('://') || !/^\p{L}*$/u.test(value)).map(({ value }) => value);
}

/** restore puts the values back into the NAME a model asked for, so it is the
 *  name on the page again. What it asks to type stays a mark, because a comment
 *  on the page could otherwise have the password typed into a field. Only what
 *  the task itself says is put back there: "Shorten https://x.test/?from=mail"
 *  asks for just that. A password or a key it says goes nowhere but into a field
 *  that is for one. The reason stays as it is, because that is written down. */
function restore(answer: string, hidden: readonly string[], secret: ReadonlySet<string>, task: string, prompt: string): string {
  const back = (part: string, may: (value: string) => boolean, plain = false) =>
    // Last first, because a later value can hold the mark of an earlier one.
    hidden.reduceRight((text, value, n) => (may(value)
      ? text.replaceAll(`[hidden-${n + 1}]`, () => (plain ? value : JSON.stringify(value).slice(1, -1))) : text), part);
  const all = (value: string) => back(value, () => true, true);
  const field = all(/"target"\s*:\s*"((?:[^"\\]|\\.)*)"/.exec(answer)?.[1] ?? '');
  const forSecrets = SECRET_FIELD.test(field) || prompt.includes(`\n- ${field} (password)`);
  // Restore evidence for comparison only. The report hides it again.
  return answer
    .replace(/"quotes?"\s*:\s*(?:"(?:[^"\\]|\\.)*"|\[\s*(?:"(?:[^"\\]|\\.)*"\s*(?:,\s*)?)*\])/g, (quote) => back(quote, () => true))
    .replace(/"target"\s*:\s*"(?:[^"\\]|\\.)*"/g, (target) => back(target, () => true))
    .replace(/"value"\s*:\s*"(?:[^"\\]|\\.)*"/g, (typed) => {
      const open = forSecrets || (all(typed).includes('://') && ADDRESS_FIELD.test(field));
      const kept = (value: string) => [value, ...hidden.filter((h, n) => value.includes(`[hidden-${n + 1}]`))].some((v) => secret.has(v));
      return back(typed, (value) => task.includes(all(value)) && (open || !kept(value)));
    });
}

/** wellFormed replaces half of a character, which cannot be encoded. */
function wellFormed(text: string): string {
  return text.replace(/[\uD800-\uDFFF]/gu, '\uFFFD');
}
