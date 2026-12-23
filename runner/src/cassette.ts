// Model answers, recorded once and replayed after.
//
// The problem this solves is not cost, though it solves that too. It is that a
// model is the only part of a run that is not deterministic, so a suite that
// asks one is a suite whose result can change with nothing in the repository
// changing. That is fine when a person is watching. It is not fine for a check
// that runs on every pull request and on a schedule, where a workflow that
// passes four times and fails the fifth teaches everybody to press re-run.
//
// So the run happens once, against a real model, and every request and answer
// is written to a directory. Every run after that reads from it. The pipeline
// is then exactly reproducible and costs nothing, and the recording is a file
// in the repository that a person can read and a reviewer can object to.
//
// The one rule that makes this safe: a replay that finds no recording does not
// quietly call the model. It fails, and the run is `blocked` rather than
// `failed`, because a missing recording is a fact about the recording and not
// about the application. A cassette that silently falls back to the network is
// a cassette that costs money on a schedule and nobody notices until the bill.

import { createHash } from 'node:crypto';
import { mkdirSync, readFileSync, writeFileSync, existsSync, readdirSync } from 'node:fs';
import { join } from 'node:path';
import type { Complete, Completion, ModelConfig } from './model.ts';
import type { CallUsage } from './usage.ts';

/** How a cassette is used. */
export type CassetteMode = 'record' | 'replay';

/** One recorded exchange, as it sits on disk. */
export interface Recording {
  /** Which model answered. Part of the key: two models given the same page do
   *  not give the same answer, and replaying one as the other is a lie. */
  readonly model: string;
  readonly provider: string;
  /** The prompt, in full. Kept so that a person reviewing the directory can
   *  see what was asked, and so a stale recording is recognisable as stale. */
  readonly prompt: string;
  readonly response: string;
  /** What this answer cost to produce, when the recording says. Older
   *  recordings predate usage and have none: replaying one counts as an
   *  unreported call rather than as a free call. */
  readonly usage?: CallUsage;
  readonly recordedAt: string;
}

export class CassetteMiss extends Error {
  constructor(key: string, dir: string, recordings: number) {
    super(
      `No recorded answer for this page (${key.slice(0, 12)}). The cassette at ${dir} holds ` +
        `${recordings} recordings and none of them matches. Either the application changed what ` +
        `the page says, a workflow was added since the cassette was made, or an older version ` +
        `recorded it and asked in other words. Re-record it with ` +
        `AF_MODEL_CASSETTE_MODE=record and a key set, and commit what changes.`,
    );
  }
}

/**
 * The key one exchange is filed under.
 *
 * The whole prompt, hashed, plus the model. The prompt already contains the
 * page's accessibility snapshot, the workflow, and the history, which is
 * everything the answer depends on. Hashing a subset would make two different
 * situations share a recording, which is worse than a miss: a miss says so and
 * a wrong hit looks like a pass.
 */
export function keyFor(prompt: string, config: ModelConfig): string {
  // The separator is a NUL, because no provider name, model name or prompt can
  // contain one, so no two different triples can hash to the same bytes. It is
  // written as an escape rather than as the character itself, and that is not a
  // style preference. The literal byte made this file BINARY to git and to
  // every text tool in the repository: `git grep -I`, tools/prosecheck,
  // tools/docs/forbidden.sh and the new tools/defercheck all skip a file
  // holding a NUL, so this source was invisible to all of them at once and
  // nothing said so. The escape produces the identical byte at run time, which
  // is why every recorded cassette key is unchanged.
  return createHash('sha256')
    .update(config.provider)
    .update('\u0000')
    .update(config.model)
    .update('\u0000')
    .update(prompt)
    .digest('hex');
}

/** Reads and writes a directory of recordings. */
export class Cassette {
  readonly #dir: string;
  readonly #mode: CassetteMode;
  /** Calls to the model that have started and not yet answered, by key. A
   *  second caller for the same key waits on the first instead of asking again,
   *  so two identical pages in flight at once are one question. Per instance and
   *  never module level: two cassettes do not share a question. */
  readonly #inFlight = new Map<string, Promise<Completion>>();
  #written = 0;
  #read = 0;

  constructor(dir: string, mode: CassetteMode) {
    this.#dir = dir;
    this.#mode = mode;
    if (mode === 'record') mkdirSync(dir, { recursive: true });
  }

  get dir(): string {
    return this.#dir;
  }
  get mode(): CassetteMode {
    return this.#mode;
  }
  /** How many exchanges this run wrote, for the line at the end. */
  get written(): number {
    return this.#written;
  }
  /** How many it replayed. Zero on a replay run means the cassette was never
   *  consulted, which is worth saying out loud: it usually means the model was
   *  not configured at all and the deterministic planner did the work. */
  get read(): number {
    return this.#read;
  }

  /** How many recordings are on disk. */
  size(): number {
    if (!existsSync(this.#dir)) return 0;
    return readdirSync(this.#dir).filter((f) => f.endsWith('.json')).length;
  }

  /**
   * Wraps a `Complete` so it records or replays.
   *
   * In record mode a hit is still served from disk rather than re-asked. Two
   * identical pages in one run are the same question, and asking twice costs
   * twice and can answer differently, which would put two answers under one
   * key.
   */
  wrap(complete: Complete): Complete {
    return async (prompt, config) => {
      const key = keyFor(prompt, config);
      const path = join(this.#dir, `${key}.json`);

      if (existsSync(path)) {
        const recorded = JSON.parse(readFileSync(path, 'utf8')) as Recording;
        this.#read += 1;
        // A hit is served from disk in either mode. In record mode two
        // identical pages are still one question, asked once; serving the
        // recording keeps the run reproducible and free. A recording never
        // asks the network, which is the whole point of replay.
        return {
          text: recorded.response,
          ...(recorded.usage === undefined ? {} : { usage: recorded.usage }),
          from: 'cassette',
        };
      }

      if (this.#mode === 'replay') throw new CassetteMiss(key, this.#dir, this.size());

      // The same question already on its way: wait for its answer rather than
      // asking again. Without this, two workers in one record run both miss the
      // file, both pay for an answer, and the later write puts a different
      // answer under a key the first one already filed.
      //
      // The waiter gets the text and a usage of zero. Its cost was counted once,
      // on the call that made it; repeating the figure would count it twice, and
      // leaving it out would read as a call the provider failed to report.
      const pending = this.#inFlight.get(key);
      if (pending) {
        const shared = await pending;
        return { text: shared.text, usage: { inputTokens: 0, outputTokens: 0 }, from: 'cassette' };
      }

      const call = this.#record(complete, prompt, config, path);
      this.#inFlight.set(key, call);
      try {
        return await call;
      } finally {
        this.#inFlight.delete(key);
      }
    };
  }

  /** Asks the provider once, writes the recording, and returns the answer. */
  async #record(
    complete: Complete, prompt: string, config: ModelConfig, path: string,
  ): Promise<Completion> {
    const completed = await complete(prompt, config);
    const text = typeof completed === 'string' ? completed : completed.text;
    const usage = typeof completed === 'string' ? undefined : completed.usage;
    const recording: Recording = {
      model: config.model,
      provider: config.provider,
      prompt,
      response: text,
      ...(usage === undefined ? {} : { usage }),
      recordedAt: new Date().toISOString(),
    };
    // Two spaces and a trailing newline, because these are committed and a
    // diff of them is meant to be readable.
    writeFileSync(path, `${JSON.stringify(recording, null, 2)}\n`);
    this.#written += 1;
    // A new recording was just produced by the provider itself, so it
    // carries from: 'provider'; a hit above carries from: 'cassette'.
    return {
      text,
      ...(usage === undefined ? {} : { usage }),
      from: 'provider',
    };
  }
}

/**
 * A cassette from the environment, or nothing.
 *
 * Two variables rather than one, and both are needed. A directory alone would
 * make record and replay the same flag, which is how a scheduled job quietly
 * re-records itself against a live model every night.
 */
export function cassetteFromEnvironment(
  env: Record<string, string | undefined>,
): Cassette | undefined {
  const dir = env.AF_MODEL_CASSETTE;
  if (!dir) return undefined;
  const mode = env.AF_MODEL_CASSETTE_MODE ?? 'replay';
  if (mode !== 'record' && mode !== 'replay') {
    throw new Error(
      `AF_MODEL_CASSETTE_MODE is "${mode}"; it is "record" or "replay". Defaulting would mean ` +
        `guessing between spending money and not running, so this stops instead.`,
    );
  }
  return new Cassette(dir, mode);
}
