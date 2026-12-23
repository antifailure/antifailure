// The credentials inside a session.
//
// A session is a few cookies or storage entries, and the token is rarely the
// whole of one: it is a field of a JSON document that is URL encoded, or base64
// behind the word "base64-", or cut over two cookies. A page that shows the
// token shows the field and not the cookie, so the field is what has to be known.

import { looksMinted } from './observe.ts';
import type { SessionItem } from './inbox.ts';

const DEEP = 8;
const MANY = 500;

const NAMED = /token|secret|key|password|session|code|jwt|credential|nonce|verifier/i;

/** sessionSecrets lists every value of a session, and every credential in it. */
export function sessionSecrets(items: readonly SessionItem[]): string[] {
  const out = new Set(items.map((item) => item.value));
  // A cookie that is too long is written as name.0, name.1 and so on.
  const cut = new Map<string, { at: number; value: string }[]>();
  for (const { name, value } of items) {
    const part = /^(.*)\.(\d+)$/.exec(name);
    if (part) cut.set(part[1]!, [...(cut.get(part[1]!) ?? []), { at: Number(part[2]), value }]);
  }
  const whole = [...cut.values()].map((parts) => parts.sort((a, b) => a.at - b.at).map((p) => p.value).join(''));
  for (const value of [...items.map((i) => i.value), ...whole]) collect(value, '', 0, out);
  return [...out];
}

function collect(value: unknown, name: string, depth: number, out: Set<string>): void {
  if (depth > DEEP || out.size > MANY) return;
  if (Array.isArray(value)) {
    for (const v of value) collect(v, name, depth + 1, out);
  } else if (value !== null && typeof value === 'object') {
    for (const [k, v] of Object.entries(value)) collect(v, k, depth + 1, out);
  } else if (typeof value === 'string') {
    const inside = opened(value);
    if (inside !== undefined) collect(inside, name, depth + 1, out);
    else if (isCredential(value, name)) out.add(value);
  }
}

/** opened takes one wrapping off a value, or nothing when there is none. */
function opened(value: string): unknown {
  if (/^\s*["[{]/.test(value)) {
    try {
      return JSON.parse(value) as unknown;
    } catch {
      return undefined;
    }
  }
  if (/%[0-9a-f]{2}/i.test(value)) {
    try {
      return decodeURIComponent(value);
    } catch {
      return undefined;
    }
  }
  // eyJ and W3 are how {" and [" begin in base64. A token of three parts begins
  // the same way and is a credential as it is.
  const encoded = /^(?:base64-)?((?:eyJ|W3|WyJ)[A-Za-z0-9+/_-]+=*)$/.exec(value)?.[1];
  return encoded === undefined ? undefined : opened(Buffer.from(encoded, 'base64').toString('utf8'));
}

/** isCredential is a string that was made and not written. */
function isCredential(value: string, name: string): boolean {
  if (/\s/.test(value) || value.length < 6) return false;
  if (/^\d{4}-\d\d-\d\d|@|^https?:/.test(value)) return false;
  if (looksMinted(value) || NAMED.test(name)) return true;
  return value.length >= 8 && /\d/.test(value) && /[A-Za-z]/.test(value);
}
