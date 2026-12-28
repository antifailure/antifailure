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
 *  them, because a sign in mints values the runner never sees in advance.
 *  Wrapping punctuation is not part of the shape: leading and trailing
 *  non-alphanumeric characters are stripped first, so a value wrapped in
 *  brackets or quotes is still minted, and a route word wrapped in them is still
 *  a route word. */
export function looksMinted(text: string): boolean {
  const decoded = decodeSegment(text);
  return [text, trimNonAlnum(text), decoded, trimNonAlnum(decoded)].some((form) => mintedShape(form));
}

/** mintedShape is whether text, as given, is a UUID, a long hex run, a JWT, a
 *  run of six or more digits, or a run of twenty or more characters that mixes
 *  letters and digits. looksMinted runs it on each form of a segment. */
function mintedShape(text: string): boolean {
  if (UUID.test(text) || HEX16.test(text) || JWT.test(text) || DIGITS6.test(text)) return true;
  return text.length >= 20 && /[A-Za-z]/.test(text) && /\d/.test(text);
}

/** namesSomebody is what an email address, a handle or a full name puts into an address:
 *  an at sign, a comma or a space, as written or escaped, and escaped again when the
 *  address is part of another. It must agree with namesSomebody in
 *  engine/internal/urlshape. */
const namesSomebody = (segment: string): boolean => /[@, ]|%(?:25)*(?:40|2c|20)/i.test(segment);

/** PLAIN_NAME is a parameter as a program calls it. Any other can hold a value. */
const PLAIN_NAME = /^[A-Za-z0-9_-]+$/;

/** trimNonAlnum strips leading and trailing characters that are not ASCII
 *  letters or digits, the wrapping punctuation looksMinted ignores. */
function trimNonAlnum(text: string): string {
  return text.replace(/^[^A-Za-z0-9]+|[^A-Za-z0-9]+$/g, '');
}

/** decodeSegment percent-decodes a segment, or returns it as it is when it
 *  cannot be decoded, the same fallback the engine's url.PathUnescape takes. */
function decodeSegment(text: string): string {
  try {
    return decodeURIComponent(text);
  } catch {
    return text;
  }
}

/** tolerantDecode percent-decodes every run of escapes at the byte level, so an
 *  invalid byte becomes U+FFFD and the valid escapes around it still decode. One
 *  bad escape or one bad byte cannot stop the rest of the text from being read. */
function tolerantDecode(text: string): string {
  const decoder = new TextDecoder('utf-8', { ignoreBOM: true });
  return text.replace(/(?:%[0-9a-fA-F]{2})+/g, (run) => {
    const bytes = Uint8Array.from((run.match(/%[0-9a-fA-F]{2}/g) ?? []).map((h) => parseInt(h.slice(1), 16)));
    return decoder.decode(bytes);
  });
}

/** secretHaystacks are the readings of text a secret is looked for in, lower
 *  cased: as written, decoded once, twice and three times (a value escaped more
 *  than once), and each of those with a plus read as a space, which is how a
 *  form encodes a space in a query. */
function secretHaystacks(text: string): string[] {
  const out = new Set<string>();
  let current = text;
  for (let depth = 0; depth < 4; depth += 1) {
    out.add(current.toLowerCase());
    out.add(current.replace(/\+/g, ' ').toLowerCase());
    const next = tolerantDecode(current);
    if (next === current) break;
    current = next;
  }
  return [...out];
}

/** strictEncode is encodeURIComponent with the characters it leaves alone,
 *  ! ' ( ) and *, also percent encoded. A server may escape a secret this way,
 *  so the secret is matched in this form too. */
function strictEncode(text: string): string {
  return encodeURIComponent(text).replace(/[!'()*]/g, (c) => `%${c.charCodeAt(0).toString(16).toUpperCase()}`);
}

/** stripTrailing removes the trailing run of TRAILING_CHARS from a secret. A
 *  secret that ends in a sentence's punctuation is also matched without it,
 *  because the address it sits in may have had that punctuation cut off. */
function stripTrailing(secret: string): string {
  let end = secret.length;
  while (end > 0 && TRAILING_CHARS.includes(secret.charAt(end - 1))) end -= 1;
  return secret.slice(0, end);
}

/** containsSecret is whether text holds a secret, in its raw form, its
 *  encodeURIComponent form or its strict form, matched case insensitively. Text
 *  is checked both as written and decoded, so a secret that was escaped into a
 *  path still matches. Each secret is also tried with its trailing punctuation
 *  removed, if at least MIN_SECRET characters remain. */
export function containsSecret(text: string, secrets: readonly string[]): boolean {
  const haystacks = secretHaystacks(text);
  for (const secret of secrets) {
    for (const candidate of [secret, stripTrailing(secret)]) {
      if (candidate.length < MIN_SECRET) continue;
      const forms = [candidate, encodeURIComponent(candidate), strictEncode(candidate)].map((f) => f.toLowerCase());
      for (const hay of haystacks) {
        if (forms.some((form) => hay.includes(form))) return true;
      }
    }
  }
  return false;
}

/** containsRedacted is whether text holds the secret marker, in its raw form,
 *  in its percent encoded form, or after decoding, matched case
 *  insensitively. A path segment or a parameter name that holds it becomes
 *  ":token" whole. */
function containsRedacted(text: string): boolean {
  const mark = SECRET_MARK.toLowerCase()
  const encoded = encodeURIComponent(SECRET_MARK).toLowerCase()
  let decoded = text
  try {
    decoded = decodeURIComponent(text)
  } catch {
    decoded = text
  }
  const haystacks = [text.toLowerCase(), decoded.toLowerCase()]
  for (const hay of haystacks) {
    if (hay.includes(mark) || hay.includes(encoded)) return true
  }
  return false;
}

/** The address every relative input is read against. It only exists so that
 *  URL can parse a path; nothing from it is kept. */
const PLACEHOLDER_BASE = 'http://placeholder.invalid';

/** reduceURL is the one form of a URL or path a report is allowed to keep.
 *
 * Only the path and the parameter NAMES survive, whether the input was absolute
 * or relative. The scheme, host and port are dropped too, because a host can
 * itself be sensitive: a per tenant subdomain, or a signed storage host whose
 * name is the credential. A non web absolute address (mailto:, data:,
 * javascript:) reduces to nothing, since it has no path worth keeping and its
 * body can hold anything. Each path segment that holds a secret, or looks
 * minted, becomes ":token". The query keeps its parameter NAMES only, first seen
 * order, each once, rendered "name=", so the shape of a request survives and no
 * value does. The fragment is never kept, because a fragment is where single page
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
  if (absolute !== undefined && absolute.protocol !== 'http:' && absolute.protocol !== 'https:') {
    return '';
  }
  let u: URL;
  try {
    u = absolute ?? new URL(raw, PLACEHOLDER_BASE);
  } catch {
    return '';
  }

  // A secret that spans pieces is broken up by the reduction below. So, for
  // each secret on its own, the pieces that hold it whole are set aside (they
  // get the usual treatment below: :token, or dropped) and what remains of the
  // address as it came in is checked again. A match left over spans pieces, or
  // sits in a piece and also across pieces, and the whole address is replaced.
  if (secrets.some((secret) => spansPieces(u, secret))) return SECRET_MARK;

  const path = u.pathname
    .split('/')
    .map((segment) =>
      looksMinted(segment) || containsSecret(segment, secrets) || containsRedacted(segment) || namesSomebody(segment) ? ':token' : segment
    )
    .join('/');

  const names: string[] = [];
  const seen = new Set<string>();
  for (const name of [...u.searchParams.keys()]) {
    if (name === '') continue;
    const rendered =
      looksMinted(name) || containsSecret(name, secrets) || containsRedacted(name) || !PLAIN_NAME.test(name)
        ? ':token'
        : encodeURIComponent(name);
    if (seen.has(rendered)) continue;
    seen.add(rendered);
    names.push(`${rendered}=`);
  }
  const query = names.length > 0 ? `?${names.join('&')}` : '';
  // Fail closed: the reduced address is checked once more.
  const reduced = `${path}${query}`;
  return containsSecret(reduced, secrets) ? SECRET_MARK : reduced;
}

/** spansPieces is whether one secret is in the address as it came in somewhere
 *  other than inside a single path segment, parameter name, parameter value or
 *  the fragment. */
function spansPieces(u: URL, secret: string): boolean {
  const own = [secret];
  if (!containsSecret(`${u.pathname}${u.search}${u.hash}`, own)) return false;
  const blank = (piece: string): string => (containsSecret(piece, own) ? '\u0000' : piece);
  const path = u.pathname.split('/').map(blank).join('/');
  const query = u.search === ''
    ? ''
    : `?${u.search.slice(1).split('&').map((pair) => {
      const at = pair.indexOf('=');
      return at < 0 ? blank(pair) : `${blank(pair.slice(0, at))}=${blank(pair.slice(at + 1))}`;
    }).join('&')}`;
  return containsSecret(`${path}${query}${blank(u.hash)}`, own);
}

/** identityValues are the string values an identity holds, which are the
 *  values a run typed and so must never appear in an address it reports. */
export function identityValues(identity: object): string[] {
  return Object.values(identity).filter((v): v is string => typeof v === 'string' && v !== '');
}

/** A URL-looking token in free text: an absolute http or https address, or a
 *  path that starts with a slash. A path is matched with or without a query,
 *  because a minted segment in a bare path ("/v/<token>") is as much a value as
 *  one in a query. A token ends at a space, a quote or an angle bracket, so a
 *  URL inside a sentence is found without taking the sentence with it.
 *  engine/internal/urlshape ScrubText matches the same shape, and the scrub
 *  golden table holds the two to it. */
const URL_TOKEN = /https?:\/\/[^\s"<>]+|\/[^\s"<>]*/g;

/** The replacement for a secret found in free text. Named, not blank, so a
 *  reader can see that something was removed and where. */
const SECRET_MARK = '[redacted]';

/** scrubReported is the one function every piece of free text a result reports
 *  passes through: a step, a detail, a reproduction line, a failed request, an
 *  exploration's missing note. A URL-looking token is reduced exactly as a
 *  recorded address is, so a query value, a fragment and a minted path segment
 *  leave, and every secret is then removed from what is left, matched case
 *  insensitively in its raw and its encoded form. Secrets shorter than the
 *  minimum are not removed, for the same reason reduceURL does not match them.
 *
 *  It is applied at the point a result is finalised, not where the text is
 *  written, because a secret can be minted after the text was written: a sign in
 *  adds its code and its link once it has them. Navigation keeps the raw address;
 *  only what is reported goes through here. */
export function scrubReported(text: string, secrets: readonly string[]): string {
  // Literal secrets go first. A secret that holds a slash, a question mark or a
  // hash would otherwise be split by the URL reduction and survive in pieces.
  const literal = removeSecrets(text, secrets);
  const reduced = scrubTokens(literal, secrets);
  return removeSecrets(reduced, secrets);
}

/** hideCut takes out the beginning of a secret that was cut short. What a page
 *  says is clipped where it is read, and a clip that falls inside a password
 *  leaves a part of it that is no longer the password anybody looks for. */
export function hideCut(text: string, secrets: readonly string[]): string {
  let out = text;
  for (const s of secrets) for (let n = s.length - 1; n >= Math.max(4, Math.ceil(s.length / 3)); n--) out = out.replaceAll(s.slice(0, n), '[redacted]');
  return out;
}

/** hideQuoted does the same for a sentence that quotes a page: runs of space are
 *  one there, so a secret with two spaces or a line break in it reads otherwise,
 *  and a quote that begins with "..." has lost its beginning. */
export function hideQuoted(text: string, secrets: readonly string[]): string {
  let out = text;
  for (const secret of secrets) {
    const s = secret.trim().replace(/\s+/g, ' ');
    if (s.length < 4) continue;
    out = hideCut(out.replaceAll(s, '[redacted]'), [s]);
    for (let n = s.length - 1; n >= Math.max(4, Math.ceil(s.length / 3)); n--) {
      const end = s.slice(-n).trimStart();
      out = out.replaceAll(`...${end}`, '...[redacted]').replaceAll(`... ${end}`, '...[redacted]');
    }
  }
  return out;
}

/** trailingChars are the characters a URL-looking token may end with without
 *  them being part of the address: a closing quote and the punctuation a
 *  sentence may end with. They are cut off the token, the core is reduced, and
 *  the run is put back unchanged, so the result never depends on how many
 *  apostrophes appeared before the token. A closing bracket is only peeled when
 *  the text before it has no unmatched opening bracket or brace, so the secret
 *  marker [redacted] and a brace wrapped segment {482913} keep their closing
 *  character. A backtick is trailing too, so a code quoted in backticks is
 *  reduced without its closing backtick. */
const TRAILING_CHARS = "' ,.:;)]`}";

/** peelTrailing peels the trailing run of TRAILING_CHARS from token one
 *  character at a time from the end. A ']' is peeled only when the text before
 *  it has no unmatched '[' (count of '[' in the remaining text is not greater
 *  than count of ']' in it), and a '}' only when it has no unmatched '{' in the
 *  same way. All other trailing characters peel unconditionally. */
function peelTrailing(token: string): { core: string; trail: string } {
  let end = token.length;
  while (end > 0) {
    const c = token.charAt(end - 1);
    if (!TRAILING_CHARS.includes(c)) break;
    if (c === ']' || c === '}') {
      const [open, closing] = c === ']' ? ['[', ']'] : ['{', '}'];
      const remaining = token.slice(0, end - 1);
      const openCount = remaining.split(open).length - 1;
      const closeCount = remaining.split(closing).length - 1;
      if (openCount > closeCount) break;
    }
    end--;
  }
  return { core: token.slice(0, end), trail: token.slice(end) };
}

/** scrubTokens reduces every URL-looking token. A token may hold an apostrophe,
 *  as a path or a fragment can, so it is cut only at a space, a double quote or
 *  an angle bracket. The trailing run of characters that surround the address
 *  but are not part of it is cut off, the core is reduced, and the run is put
 *  back unchanged, so the quoting around an address never depends on how many
 *  apostrophes appeared before the token. */
function scrubTokens(text: string, secrets: readonly string[]): string {
  return text.replace(URL_TOKEN, (token: string) => {
    // A secret that ends in punctuation is matched in the whole token first. Peeling
    // the punctuation off would cut the secret short, so the whole token is reduced
    // and the trailing run is not put back.
    if (containsSecret(token, secrets)) return reduceURL(token, secrets);
    const { core, trail } = peelTrailing(token);
    return reduceURL(core, secrets) + trail;
  });
}

/** removeSecrets replaces every secret in text, longest first, in its raw and
 *  its percent encoded form, matched case insensitively. A secret shorter than
 *  the minimum is not a secret worth hiding, so it is skipped. */
function removeSecrets(text: string, secrets: readonly string[]): string {
  const forms = new Set<string>();
  for (const full of secrets) {
    // A secret that ends in punctuation is also removed without it, when enough
    // of it is left: all but one character of a secret is the secret.
    for (const secret of [full, stripTrailing(full)]) {
      if (secret.length < MIN_SECRET) continue;
      forms.add(secret);
      forms.add(encodeURIComponent(secret));
      forms.add(strictEncode(secret));
    }
  }
  let out = text;
  for (const form of [...forms].sort((a, b) => b.length - a.length)) {
    out = out.replace(new RegExp(escapeRegExp(form), 'gi'), SECRET_MARK);
  }
  return out;
}

function escapeRegExp(text: string): string {
  return text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

/** ReachedLog is the requests a browser session reached the application with,
 *  each method and path once, in first seen order, and at most cap of them.
 *
 *  It is its own class so a session and the fakes that stand in for one share a
 *  single implementation of the rule that matters: clear forgets what was seen,
 *  dedup set included. A request that is made again after a clear is recorded
 *  again. An index into the list cannot express that, because a request that
 *  repeats an earlier one is never appended, so the index of its first hit is
 *  the wrong place to start counting from after a sign in. */
export class ReachedLog {
  readonly #cap: number;
  readonly #items: ObservedRequest[] = [];
  readonly #seen = new Set<string>();

  constructor(cap: number) {
    this.#cap = cap;
  }

  add(method: string, path: string): void {
    const key = `${method} ${path}`;
    if (this.#seen.has(key) || this.#items.length >= this.#cap) return;
    this.#seen.add(key);
    this.#items.push({ method, path });
  }

  /** clear forgets every request so far, and the dedup keys with them. */
  clear(): void {
    this.#items.length = 0;
    this.#seen.clear();
  }

  list(): ObservedRequest[] {
    return this.#items.map((r) => ({ method: r.method, path: r.path }));
  }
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
