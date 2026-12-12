// What a workflow's run reports about where it went: the document URLs its page
// stood on, and the requests the session reached the application with.
//
// This is the observation a coverage report reads. Three things make it safe to
// report. Every value the run typed is removed from every URL and path before
// it is kept, because a form submitted with GET puts its fields in the address
// bar. Every credential the run held, and every one-time value the sign in
// minted, is removed too, along with any path segment or query name shaped like
// a token, so a magic link or an OAuth code cannot reach a report through an
// address. And each collector is owned by one run, so workflows that run at the
// same time never share a list.

/** The most document URLs one workflow reports. */
export const MAX_VISITED = 200;
/** The most distinct method and path pairs one workflow reports. */
export const MAX_REQUESTS = 500;

/** One request the application received during a workflow. */
export interface ObservedRequest {
  readonly method: string;
  readonly path: string;
}

/** What a workflow observed, in the shape the result carries. A field is
 *  absent when there is nothing to report, so an older reader and a run that
 *  observed nothing both read as no observation. */
export interface Observed {
  visited?: string[];
  requests?: ObservedRequest[];
}

/** redactTyped removes every value of an identity from a URL or a path.
 *
 * Each value is removed in its raw form and in its encodeURIComponent form,
 * because a value that was typed into a query string travels escaped. The
 * identity is whatever the run typed, so the mechanism does not depend on what
 * the value looks like. Explorer.redact uses this same function so a finding
 * and a workflow report never disagree about what was typed.
 */
export function redactTyped(identity: object, url: string): string {
  let out = url;
  for (const value of Object.values(identity)) {
    if (typeof value !== 'string' || !value) continue;
    for (const form of [value, encodeURIComponent(value)]) {
      out = out.split(form).join('[typed]');
    }
  }
  return out;
}

/** The shortest secret that is matched. A value of three characters or fewer
 *  would match a route word by accident ("ab", "123"), so it is not a secret
 *  worth hiding in a URL. */
const MIN_SECRET = 4;

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const HEX16 = /^[0-9a-f]{16,}$/i;
const JWT = /^[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}$/;
const DIGITS6 = /^\d{6,}$/;

/** looksMinted is whether a segment or a parameter name has the shape of a
 *  value an application issues rather than a word it names things with: a UUID,
 *  a long hex run, a JWT, a run of six or more digits, or a long mix of letters
 *  and digits. Those are kept out of a report whether or not the run ever held
 *  them, because a sign in mints values the runner never sees in advance. */
function looksMinted(text: string): boolean {
  if (UUID.test(text) || HEX16.test(text) || JWT.test(text) || DIGITS6.test(text)) return true;
  return text.length >= 20 && /[A-Za-z]/.test(text) && /\d/.test(text);
}

/** containsSecret is whether text holds a secret, in its raw form or in its
 *  encoded form, matched case insensitively. Text is checked both as written
 *  and decoded, so a secret that was escaped into a path still matches. */
function containsSecret(text: string, secrets: readonly string[]): boolean {
  let decoded = text;
  try {
    decoded = decodeURIComponent(text);
  } catch {
    decoded = text;
  }
  const haystacks = [text.toLowerCase(), decoded.toLowerCase()];
  for (const secret of secrets) {
    if (secret.length < MIN_SECRET) continue;
    const raw = secret.toLowerCase();
    const escaped = encodeURIComponent(secret).toLowerCase();
    for (const hay of haystacks) {
      if (hay.includes(raw) || hay.includes(escaped)) return true;
    }
  }
  return false;
}

/** The address every relative input is read against. It only exists so that
 *  URL can parse a path; nothing from it is kept. */
const PLACEHOLDER_BASE = 'http://placeholder.invalid';

/** reduceURL is the one form of a URL or path a report is allowed to keep.
 *
 * The origin stays when the input was absolute, and a relative path stays
 * relative. Each path segment that holds a secret, or looks minted, becomes
 * ":token". The query keeps its parameter NAMES only, first seen order, each
 * once, rendered "name=", so the shape of a request survives and no value does.
 * The fragment is never kept, because a fragment is where single page
 * applications put a token they have just received. Input that cannot be read
 * as a URL reduces to the empty string, which is recorded as nothing at all.
 */
export function reduceURL(raw: string, secrets: readonly string[]): string {
  if (raw === '') return '';
  let absolute: URL | undefined;
  try {
    absolute = new URL(raw);
  } catch {
    absolute = undefined;
  }
  let u: URL;
  try {
    u = absolute ?? new URL(raw, PLACEHOLDER_BASE);
  } catch {
    return '';
  }

  const origin = absolute === undefined
    ? ''
    : absolute.host ? `${absolute.protocol}//${absolute.host}` : absolute.protocol;
  const path = u.pathname
    .split('/')
    .map((segment) => (looksMinted(segment) || containsSecret(segment, secrets) ? ':token' : segment))
    .join('/');

  const names: string[] = [];
  const seen = new Set<string>();
  for (const name of [...u.searchParams.keys()]) {
    if (name === '') continue;
    const rendered = looksMinted(name) || containsSecret(name, secrets)
      ? ':token'
      : encodeURIComponent(name);
    if (seen.has(rendered)) continue;
    seen.add(rendered);
    names.push(`${rendered}=`);
  }
  const query = names.length > 0 ? `?${names.join('&')}` : '';
  return `${origin}${path}${query}`;
}

/** identityValues are the string values an identity holds, which are the
 *  values a run typed and so must never appear in an address it reports. */
export function identityValues(identity: object): string[] {
  return Object.values(identity).filter((v): v is string => typeof v === 'string' && v !== '');
}

/** Observation collects the visits and requests of one run. Give it the
 *  identity the run typed so every value is redacted as it is recorded, and the
 *  secrets the run holds so every token is reduced out of an address. Without an
 *  identity it records what it is given, which is how a run merges the results
 *  of its attempts: each attempt's values were already reduced when they were
 *  recorded.
 *
 *  The secrets array is read at the moment a URL is recorded, not copied, so a
 *  sign in can add the code and link it minted after the observation was made.
 */
export class Observation {
  readonly #identity: object | undefined;
  readonly #secrets: string[];
  readonly #visited: string[] = [];
  readonly #visitedSeen = new Set<string>();
  readonly #requests: ObservedRequest[] = [];
  readonly #requestSeen = new Set<string>();

  constructor(identity?: object, secrets: string[] = []) {
    this.#identity = identity;
    this.#secrets = secrets;
  }

  /** visit records a document URL the page stood on. An empty URL names no
   *  document, so it is not recorded. */
  visit(url: string): void {
    if (!url) return;
    this.#addVisit(this.#redact(url));
  }

  /** request records a request the application received, by method and path. */
  request(method: string, path: string): void {
    this.#addRequest(method, this.#redact(path));
  }

  /** reached records every request a session reached the application with. */
  reached(requests: readonly ObservedRequest[]): void {
    for (const r of requests) this.request(r.method, r.path);
  }

  /** merge adds what another observation holds, keeping first seen order and
   *  the same caps. The other observation is not changed. */
  merge(other: Observation): void {
    for (const url of other.#visited) this.#addVisit(url);
    for (const r of other.#requests) this.#addRequest(r.method, r.path);
  }

  /** snapshot returns what was observed, with a field omitted when empty. */
  snapshot(): Observed {
    return {
      ...(this.#visited.length > 0 ? { visited: [...this.#visited] } : {}),
      ...(this.#requests.length > 0
        ? { requests: this.#requests.map((r) => ({ method: r.method, path: r.path })) }
        : {}),
    };
  }

  #redact(text: string): string {
    const typed = this.#identity === undefined ? text : redactTyped(this.#identity, text);
    const typedValues = this.#identity === undefined ? [] : identityValues(this.#identity);
    return reduceURL(typed, [...typedValues, ...this.#secrets]);
  }

  #addVisit(url: string): void {
    if (url === '' || this.#visitedSeen.has(url) || this.#visited.length >= MAX_VISITED) return;
    this.#visitedSeen.add(url);
    this.#visited.push(url);
  }

  #addRequest(method: string, path: string): void {
    if (path === '') return;
    const key = `${method} ${path}`;
    if (this.#requestSeen.has(key) || this.#requests.length >= MAX_REQUESTS) return;
    this.#requestSeen.add(key);
    this.#requests.push({ method, path });
  }
}
