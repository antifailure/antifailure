// What a workflow's run reports about where it went: the document URLs its page
// stood on, and the requests the session reached the application with.
//
// This is the observation a coverage report reads. Two things make it safe to
// report. Every value the run typed is removed from every URL and path before
// it is kept, because a form submitted with GET puts its fields in the address
// bar. And each collector is owned by one run, so workflows that run at the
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

/** Observation collects the visits and requests of one run. Give it the
 *  identity the run typed so every value is redacted as it is recorded. Without
 *  one it records exactly what it is given, which is how a run merges the
 *  results of its attempts: each attempt's values were already redacted with
 *  that attempt's own identity. */
export class Observation {
  readonly #identity: object | undefined;
  readonly #visited: string[] = [];
  readonly #visitedSeen = new Set<string>();
  readonly #requests: ObservedRequest[] = [];
  readonly #requestSeen = new Set<string>();

  constructor(identity?: object) {
    this.#identity = identity;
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
    return this.#identity === undefined ? text : redactTyped(this.#identity, text);
  }

  #addVisit(url: string): void {
    if (this.#visitedSeen.has(url) || this.#visited.length >= MAX_VISITED) return;
    this.#visitedSeen.add(url);
    this.#visited.push(url);
  }

  #addRequest(method: string, path: string): void {
    const key = `${method} ${path}`;
    if (this.#requestSeen.has(key) || this.#requests.length >= MAX_REQUESTS) return;
    this.#requestSeen.add(key);
    this.#requests.push({ method, path });
  }
}
