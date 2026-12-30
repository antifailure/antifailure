// The inbox is how an agent gets past a sign in it did not set up.
//
// A workflow that says "sign up and confirm your email" is waiting on a
// message nobody will deliver, because the environment captured it instead.
// This reads it back, and it waits by polling rather than by sleeping: a
// fixed sleep is either too short on a slow machine or wasted on a fast one,
// and a suite of thirty workflows pays that cost thirty times.

import { setTimeout as delay } from 'node:timers/promises';

/** One captured message. */
export interface Message {
  readonly seq: number;
  readonly at: string;
  readonly provider: string;
  readonly kind: string;
  readonly from?: string;
  readonly to?: readonly string[];
  readonly subject?: string;
  readonly text?: string;
  readonly html?: string;
  readonly links?: readonly string[];
  /** The link most likely to be the one the workflow needs. */
  readonly link?: string;
  /** A one time code found in the body. */
  readonly code?: string;
}

/** One item in a session bundle. */
export interface SessionItem {
  readonly kind: 'cookie' | 'local_storage';
  readonly name: string;
  readonly value: string;
}

/** A session bundle returned by the environment for a persona that signs in with login: session. */
export interface SessionBundle {
  readonly storage: 'cookie' | 'local_storage';
  readonly items: readonly SessionItem[];
}

/** What to wait for. */
export interface Match {
  readonly to?: string;
  readonly subjectContains?: string;
  /** hasLink waits for a message carrying a link, which is what a magic link
   *  flow needs and what an announcement email does not have. */
  readonly hasLink?: boolean;
  readonly hasCode?: boolean;
}

/** Reads what the environment captured. */
export interface InboxSource {
  list(limit: number): Promise<readonly Message[]>;
  /** Returns the newest code for a recipient issued after a sequence number.
   *  The engine's answer to "give me the newest code for this recipient issued after this sequence number",
   *  which may make one on demand (once, honoring the cooldown) for a persona that signs in by mail. */
  issue?(to: string, since: number, timeoutMs: number): Promise<Message>;
  /** Returns a session bundle for a persona whose login is 'session'.
   *  Prints a session bundle: JSON {"storage":"cookie"|"local_storage","items":[{"kind":"cookie"|"local_storage","name":"...","value":"..."}]}. */
  session?(persona: string): Promise<SessionBundle>;
}

/** matches reports whether a message is the one being waited for. */
export function matches(message: Message, want: Match): boolean {
  if (want.to) {
    const to = message.to ?? [];
    if (!to.some((r) => r.toLowerCase() === want.to!.toLowerCase())) return false;
  }
  if (want.subjectContains) {
    const subject = (message.subject ?? '').toLowerCase();
    if (!subject.includes(want.subjectContains.toLowerCase())) return false;
  }
  if (want.hasLink && !message.link) return false;
  if (want.hasCode && !message.code) return false;
  return true;
}

/** waitFor blocks until a matching message arrives.
 *
 * It checks what already arrived before waiting, and that order is the whole
 * correctness of it. The message is usually sent before anybody starts waiting
 * for it, so a wait that only looks forward passes on a slow machine and fails
 * on a fast one, which is the definition of a flaky test.
 */
export async function waitFor(
  source: InboxSource,
  want: Match,
  options: { timeoutMs?: number; intervalMs?: number; after?: number } = {},
): Promise<Message> {
  const timeoutMs = options.timeoutMs ?? 30_000;
  const intervalMs = options.intervalMs ?? 250;
  const after = options.after ?? 0;
  const deadline = Date.now() + timeoutMs;

  for (;;) {
    const messages = await source.list(200);
    // Newest first, because a flow that sends two of the same message wants
    // the one it just triggered rather than the one from the last run.
    const found = [...messages]
      .filter((m) => m.seq > after)
      .sort((a, b) => b.seq - a.seq)
      .find((m) => matches(m, want));
    if (found) return found;

    if (Date.now() >= deadline) {
      throw new InboxTimeout(want, messages);
    }
    await delay(intervalMs);
  }
}

/** The stand in the engine prints for a code, link or body when it is not told
 *  to reveal them. Typed into a sign in form it would fail every sign in with
 *  no hint why, so a message that carries it is refused outright. */
export const REDACTED = '[redacted]';
const REDACTED_MESSAGE =
  'The engine printed the sign in values as "[redacted]". The runner asks for them with --reveal, ' +
  'so this engine is not honoring it, or is older or newer than the runner expects.';

/** isRedacted reports whether a message carries the engine's redaction stand in. */
export function isRedacted(m: Message): boolean {
  return m.code === REDACTED || m.link === REDACTED || m.text === REDACTED || m.html === REDACTED
    || (m.links ?? []).includes(REDACTED);
}

/** EngineOutputError is thrown when the engine's command output cannot be
 * parsed or has an unexpected shape. Its message is fixed and contains no
 * part of the engine's output, because that output can hold codes, tokens,
 * or keys. No cause is attached.
 */
export class EngineOutputError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'EngineOutputError';
  }
}

/** InboxTimeout says what was waited for and what did arrive.
 *
 * Listing what did arrive is the difference between "no message came" and a
 * diagnosis: nine times out of ten the message is there and addressed to a
 * different persona, or the subject is not what the workflow assumed.
 */
export class InboxTimeout extends Error {
  readonly want: Match;
  readonly arrived: readonly Message[];

  constructor(want: Match, arrived: readonly Message[]) {
    const described = describeMatch(want);
    const summary = arrived.length === 0
      ? 'Nothing was captured at all.'
      : `What did arrive: ${arrived
          .slice(-5)
          .map((m) => `${(m.to ?? []).join(', ')} "${m.subject ?? ''}"`)
          .join('; ')}.`;
    super(`No message matching ${described} arrived. ${summary}`);
    this.name = 'InboxTimeout';
    this.want = want;
    this.arrived = arrived;
  }
}

function describeMatch(want: Match): string {
  const parts: string[] = [];
  if (want.to) parts.push(`to ${want.to}`);
  if (want.subjectContains) parts.push(`with "${want.subjectContains}" in the subject`);
  if (want.hasLink) parts.push('carrying a link');
  if (want.hasCode) parts.push('carrying a code');
  return parts.length > 0 ? parts.join(' ') : 'anything';
}

/** engineArguments is one engine command as the runner sends it: the command,
 *  and the environment it is about.
 *
 *  Told nothing, the engine reads the branch that is checked out in the
 *  directory it runs in. That is the wrong environment for the baseline the
 *  security check brings up beside the one under test, which is driven from
 *  the same directory under a branch name of its own, and for a run that was
 *  given a branch other than the one checked out.
 *  The runner pressed sign in on the baseline's page, the link was captured in
 *  the baseline's inbox, and the wait below looked in the candidate's inbox
 *  for thirty seconds and gave up, for every sign in that reads a link or a
 *  code. A persona that signs in with a session was handed one minted for the
 *  candidate. The baseline was then compared as an application nobody had
 *  signed in to.
 *
 *  One argument rather than a flag and a value, so a branch whose name begins
 *  with a dash is still a name.
 */
export function engineArguments(args: readonly string[], branch: string | undefined): string[] {
  return branch ? [...args, `--branch=${branch}`] : [...args];
}

/** How the engine binary is run. main.ts hands over execFile; a test hands
 *  over something that writes down what it was asked. */
export type EngineExec = (
  file: string,
  args: readonly string[],
  options: { readonly cwd: string; readonly maxBuffer: number },
) => Promise<{ readonly stdout: string }>;

/** engineInbox is the inbox of the environment a job drives, read through the
 *  engine that sent the job. Every command it sends names the job's branch. */
export function engineInbox(
  af: string,
  job: { readonly work_dir?: string; readonly branch?: string },
  exec: EngineExec,
): CommandInbox {
  const cwd = job.work_dir ?? process.cwd();
  return new CommandInbox(async (args) => {
    const { stdout } = await exec(af, engineArguments(args, job.branch), {
      cwd,
      maxBuffer: 32 * 1024 * 1024,
    });
    return stdout;
  });
}

/** noMessageCame reports whether `af inbox wait` ended because the time was over. It
 *  prints its error as a document, and only the code is read, because the rest can quote
 *  what the environment holds. */
function noMessageCame(err: unknown): boolean {
  const out = (err as { stdout?: unknown } | null)?.stdout;
  if (typeof out !== 'string') return false;
  try {
    return (JSON.parse(out) as { code?: unknown } | null)?.code === 'AF-NET-011';
  } catch {
    return false;
  }
}

function count(n: number, thing: string): string {
  return `${n} ${thing}${n === 1 ? '' : 's'}`;
}

/** CommandInbox reads the inbox through the engine's own command.
 *
 * Going through af rather than talking to the sidecar directly means the
 * runner does not need to know where the environment is, and the two cannot
 * disagree about what a captured message looks like.
 */
export class CommandInbox implements InboxSource {
  readonly #run: (args: readonly string[]) => Promise<string>;

  // Written out rather than as a parameter property, because the runner has no
  // build step: Node runs the TypeScript directly by stripping the types, and
  // stripping cannot rewrite a parameter property into an assignment. The same
  // rules out enums and namespaces. The cost is a line; the saving is an
  // entire toolchain between the source and what runs.
  constructor(run: (args: readonly string[]) => Promise<string>) {
    this.#run = run;
  }

  async list(limit: number): Promise<readonly Message[]> {
    let out: string;
    try {
      out = await this.#run(['inbox', 'list', '--limit', String(limit), '--reveal', '-o', 'json']);
    } catch {
      throw new EngineOutputError('The engine could not be asked for the inbox.');
    }
    let parsed: unknown;
    try {
      parsed = JSON.parse(out || '[]');
    } catch {
      throw new EngineOutputError('The engine returned an inbox listing in a shape the runner does not know.');
    }
    const list = Array.isArray(parsed) ? (parsed as Message[]) : [];
    if (list.some(isRedacted)) throw new EngineOutputError(REDACTED_MESSAGE);
    return list;
  }

  async issue(to: string, since: number, timeoutMs: number): Promise<Message> {
    const timeoutSec = Math.max(1, Math.ceil(timeoutMs / 1000));
    const args = ['inbox', 'wait', '--to', to, '--since', String(since), '--timeout', `${timeoutSec}s`, '--reveal', '-o', 'json'];
    let out: string;
    try {
      out = await this.#run(args);
    } catch (err) {
      if (!noMessageCame(err)) throw new EngineOutputError('The engine could not be asked for a sign in code.');
      throw new EngineOutputError(await this.#whatCame(to, since, timeoutSec));
    }
    let parsed: unknown;
    try {
      parsed = JSON.parse(out);
    } catch {
      throw new EngineOutputError('The engine returned a message in a shape the runner does not know.');
    }
    if (!parsed || typeof parsed !== 'object' || !('seq' in parsed) || typeof (parsed as Record<string, unknown>).seq !== 'number') {
      throw new EngineOutputError('The engine returned a message in a shape the runner does not know.');
    }
    if (isRedacted(parsed as Message)) throw new EngineOutputError(REDACTED_MESSAGE);
    return parsed as Message;
  }

  /** #whatCame says that the application sent nothing to sign in with, and how many other
   *  messages it sent. Only counts: a subject often holds the code itself. */
  async #whatCame(to: string, since: number, seconds: number): Promise<string> {
    const nothing = `No message with a code or a link reached ${to} within ${count(seconds, 'second')} ` +
      'after the page was asked to send one.';
    let later: readonly Message[];
    try {
      later = (await this.list(200)).filter((m) => m.seq > since);
    } catch {
      return nothing;
    }
    if (later.length === 0) return `${nothing} The application sent no message at all in that time.`;
    const same = later.filter((m) => matches(m, { to })).length;
    const other = later.length - same;
    const said = [
      ...(same > 0 ? [`${count(same, 'message')} to this address without a code or a link`] : []),
      ...(other > 0 ? [`${count(other, 'message')} to other addresses`] : []),
    ];
    return `${nothing} The application did send ${said.join(' and ')}.`;
  }

  async session(persona: string): Promise<SessionBundle> {
    let out: string;
    try {
      out = await this.#run(['personas', 'session', persona, '-o', 'json']);
    } catch {
      throw new EngineOutputError('The engine could not be asked for a session.');
    }
    let parsed: unknown;
    try {
      parsed = JSON.parse(out);
    } catch {
      throw new EngineOutputError('The engine returned a session in a shape the runner does not know.');
    }
    if (!parsed || typeof parsed !== 'object') {
      throw new EngineOutputError('The engine returned a session in a shape the runner does not know.');
    }
    const obj = parsed as Record<string, unknown>;
    if (obj.storage !== 'cookie' && obj.storage !== 'local_storage') {
      throw new EngineOutputError('The engine returned a session in a shape the runner does not know.');
    }
    if (!Array.isArray(obj.items) || obj.items.length === 0) {
      throw new EngineOutputError('The engine returned a session in a shape the runner does not know.');
    }
    for (const item of obj.items) {
      if (!item || typeof item !== 'object') {
        throw new EngineOutputError('The engine returned a session in a shape the runner does not know.');
      }
      const itemObj = item as Record<string, unknown>;
      if (itemObj.kind !== 'cookie' && itemObj.kind !== 'local_storage') {
        throw new EngineOutputError('The engine returned a session in a shape the runner does not know.');
      }
      if (typeof itemObj.name !== 'string' || typeof itemObj.value !== 'string') {
        throw new EngineOutputError('The engine returned a session in a shape the runner does not know.');
      }
    }
    return parsed as SessionBundle;
  }
}
