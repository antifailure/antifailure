// The last step of every driver, and the only way into the result document.
//
// WHY IT IS ONE PLACE. The browser driver took secrets out of its results and
// the terminal, desktop and mobile drivers built theirs by hand and did not. A
// program that printed the password of a test user when it failed had it copied
// into the comment on the pull request. A rule each driver has to remember is
// one the next driver forgets, so ResultDocument takes `Finished` and nothing
// else, and only finish() makes one: a driver that goes around it does not
// compile.
//
// The order is clean, hide, and only then cut. A colour code, a line break or a
// cut in the middle of a secret leaves two halves that nobody looks for.

import type { WorkflowResult } from './execute.ts';
import type { LiveSink } from './live.ts';
import { hideQuoted, scrubReported } from './observe.ts';

declare const finished: unique symbol;
export type Finished = WorkflowResult & { readonly [finished]: true };

export interface Known {
  /** The values the engine keeps out of everything it writes. */
  readonly secrets: readonly string[];
  /** Secrets that are short enough to be a part of an ordinary word. They are
   *  hidden only where they stand by themselves. */
  readonly short: readonly string[];
  /** The passwords made for the test users of this run. A part of one that is
   *  left at the edge of a quote is hidden as well. */
  readonly personal: readonly string[];
}

const MARK = '[redacted]';
/** Between two steps. No program can print it into one: plain() takes it out. */
const SEAM = '\u0000';
/** Shorter than this, a value spread over spaces is found in ordinary words. */
const MIN_SPREAD = 8;

/** plain takes out what steers a terminal and is no text: colours, titles,
 *  cursor moves and the other control characters. Line ends and tabs stay. */
export function plain(text: string): string {
  return text
    // eslint-disable-next-line no-control-regex
    .replace(/(?:\u001b\]|\u009d)[^\u0007\u001b\u009c]*(?:\u0007|\u001b\\|\u009c)?/g, '')
    // eslint-disable-next-line no-control-regex
    .replace(/(?:\u001b\[|\u009b)[0-?]*[ -/]*[@-~]?/g, '')
    // eslint-disable-next-line no-control-regex
    .replace(/\u001b[ -/]*[0-~]?/g, '')
    // eslint-disable-next-line no-control-regex
    .replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f\u200b\u2060\ufeff]/g, '');
}

/** squeeze is a text without its spaces, in lower case, and where each letter
 *  that is left stood. */
function squeeze(text: string): { letters: string; at: number[] } {
  let letters = ''; const at: number[] = [];
  for (let i = 0; i < text.length; i++) {
    const c = text[i]!;
    if (c === SEAM || /\s/.test(c)) continue;
    const low = c.toLowerCase();
    letters += low.length === 1 ? low : c;
    at.push(i);
  }
  return { letters, at };
}

/** hideSpread takes out every secret, also one that a line break or the edge of
 *  a narrow screen divides. A seam inside one stays, so that steps stay apart. */
function hideSpread(text: string, secrets: readonly string[]): string {
  const { letters, at } = squeeze(text); const spans: [number, number][] = [];
  for (const secret of secrets) {
    const s = squeeze(secret).letters;
    if (s.length < MIN_SPREAD) continue;
    for (let i = letters.indexOf(s); i >= 0; i = letters.indexOf(s, i + s.length)) spans.push([at[i]!, at[i + s.length - 1]! + 1]);
  }
  if (spans.length === 0) return text;
  spans.sort((a, b) => a[0] - b[0]);
  let out = ''; let from = 0;
  for (const [start, end] of spans) {
    if (end <= from) continue;
    const begin = Math.max(start, from);
    // Two that overlap are one mark.
    out += text.slice(from, begin) + (begin === from && from > 0 && out.endsWith(MARK) ? '' : MARK) + SEAM.repeat(text.slice(begin, end).split(SEAM).length - 1);
    from = end;
  }
  return out + text.slice(from);
}

/** hideAlone takes out the short ones. */
function hideAlone(text: string, short: readonly string[]): string {
  let out = text;
  for (const s of short) out = out.replace(new RegExp(`(?<![\\p{L}\\p{N}_])${s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}(?![\\p{L}\\p{N}_])`, 'gu'), MARK);
  return out;
}

const ADDRESS_PASSWORD = /\b([a-z][a-z0-9+.-]*:\/\/[^\s:/@]*:)([^\s@/]+)(?=@)/gi;

/** hideSecrets is for text that somebody is going to quote or cut. */
export function hideSecrets(text: string, known: Known): string {
  return hideAlone(hideSpread(plain(text), [...known.secrets, ...known.personal]).replace(ADDRESS_PASSWORD, `$1${MARK}`), known.short);
}

/** hideSteps does it for texts that were one, such as the lines of an output. */
function hideSteps(steps: readonly string[], known: Known): string[] {
  if (steps.length === 0) return [];
  return hideSpread(steps.map(plain).join(SEAM), [...known.secrets, ...known.personal])
    .split(SEAM).map((s) => hideAlone(s.replace(ADDRESS_PASSWORD, `$1${MARK}`), known.short));
}

/** Every is a type with no field left out: one that may be absent has to be
 *  named all the same. */
type Every<T> = { [K in keyof Required<T>]: T[K] | undefined };
/** present drops the fields that are absent. */
function present<T extends object>(o: T): { [K in keyof T]: Exclude<T[K], undefined> } {
  return Object.fromEntries(Object.entries(o).filter(([, v]) => v !== undefined)) as never;
}

/** finish is the last step. It is safe to do twice, and the browser's results,
 *  which were finished once with the codes and links of their own sign in, are. */
export function finish(raw: WorkflowResult, known: Known): Finished {
  const all = [...known.secrets, ...known.personal];
  const scrub = (text: string) => scrubReported(text, all);
  const say = (text: string) => hideQuoted(scrub(hideSecrets(text, known)), known.personal);
  const lines = (list: readonly string[]) => hideSteps(list, known).map(scrub);
  // Every field by its name and none by spreading, so that a field added later
  // does not compile until somebody has said here what happens to it.
  const done: Every<WorkflowResult> = {
    workflow: raw.workflow,
    scheduling: raw.scheduling ? { start: raw.scheduling.start, rank: raw.scheduling.rank } : undefined,
    personality: raw.personality,
    outcome: {
      verdict: raw.outcome.verdict,
      cause: raw.outcome.cause,
      detail: say(raw.outcome.detail),
      reproduction: raw.outcome.reproduction.map(say),
      attempts: raw.outcome.attempts.map((a) => ({ cause: a.cause, detail: say(a.detail), durationMs: a.durationMs })),
    } satisfies Every<WorkflowResult['outcome']>,
    steps: lines(raw.steps),
    evidence: present({
      // Files that are opened later. The runner names them and no page does.
      video: raw.evidence.video, trace: raw.evidence.trace, screenshot: raw.evidence.screenshot,
      // Numbers, one for each step, and hiding never adds or drops a step.
      stepsAt: raw.evidence.stepsAt, failedAt: raw.evidence.failedAt,
      console: lines(raw.evidence.console), failed: lines(raw.evidence.failed),
    } satisfies Every<WorkflowResult['evidence']>),
    durationMs: raw.durationMs,
    startedAt: raw.startedAt,
    finishedAt: raw.finishedAt,
    usage: raw.usage,
    visited: raw.visited?.map(say),
    requests: raw.requests?.map((r) => ({ method: r.method, path: say(r.path) })),
    // The engine looks these hosts up in what the network refused, so they go as they
    // are. It hides what is secret in them before anything is shown or stored.
    refused: raw.refused?.map((r) => ({ host: r.host, port: r.port, kind: r.kind, needed: r.needed })),
    controlVerdicts: raw.controlVerdicts,
    controlLeaves: raw.controlLeaves?.map(leaf => ({
      labels: leaf.labels.map(say),
      status: leaf.status,
    })),
    alternatives: raw.alternatives?.map(say),
    serverErrors: raw.serverErrors?.map((e) => ({ page: say(e.page), status: e.status })),
  };
  return present(done) as Finished;
}

/** quiet is a live channel that says no secret either. A step that ends with
 *  the beginning of one waits for the next, because the other half may be the
 *  next line. */
export function quiet(sink: LiveSink, known: Known): LiveSink {
  type Step = Parameters<LiveSink['step']>[1];
  const waiting = new Map<string, Step[]>();
  const scrub = (text: string) => scrubReported(text, [...known.secrets, ...known.personal]);
  const secrets = [...known.secrets, ...known.personal].map((s) => squeeze(s).letters).filter((s) => s.length >= MIN_SPREAD);
  /** begun is how many letters at the end could be the start of a secret. */
  const begun = (letters: string, least: number) => Math.max(0, ...secrets.map((s) => { for (let n = Math.min(s.length - 1, letters.length); n >= least; n--) if (letters.endsWith(s.slice(0, n))) return n; return 0; }));
  const flush = (agent: string, over: boolean) => {
    const held = waiting.get(agent); if (!held) return;
    waiting.delete(agent);
    let joined = held.map((h) => plain(h.text)).join(SEAM);
    if (over) {
      // Nothing more comes, and what is left is half a secret.
      const { letters, at } = squeeze(joined); const n = begun(letters, MIN_SPREAD);
      if (n > 0) { const cut = at[letters.length - n]!; joined = joined.slice(0, cut) + MARK + SEAM.repeat(joined.slice(cut).split(SEAM).length - 1); }
    }
    const texts = hideSteps(joined.split(SEAM), known);
    held.forEach((h, i) => {
      const step: Every<Step> = { text: scrub(texts[i] ?? ''), url: h.url === undefined ? undefined : scrub(hideSecrets(h.url, known)), action: h.action === undefined ? undefined : hideSecrets(h.action, known) };
      sink.step(agent, present(step));
    });
  };
  // Each by its name: what is added to the channel has to be thought about here.
  return {
    hello(run) { sink.hello(run); },
    // A picture. Nothing in it can be read here, and it stays on this machine.
    frame(agent, ev) { sink.frame(agent, ev); },
    close: () => sink.close(),
    agent(desc, state, verdict) { if (state === 'ended' || state === 'error') flush(desc.id, true); sink.agent(desc, state, verdict); },
    step(agent, ev) {
      const held = [...(waiting.get(agent) ?? []), ev]; waiting.set(agent, held);
      if (begun(squeeze(held.map((h) => plain(h.text)).join(SEAM)).letters, 4) === 0) flush(agent, false);
    },
    done(counts) { for (const a of [...waiting.keys()]) flush(a, true); sink.done(counts); },
  };
}
