// What a phone or a desktop application may say in a report.
//
// An application shows, throws and logs whatever it likes, and that can be what
// somebody typed. The order is always the same: take out what nobody can see,
// take out the secrets, and only then shorten. A text that is shortened first can
// be cut through a password, and what is left of it is no longer the password
// anybody searches for.

import { clipReported } from '../browser.ts';
import { credentialsOf, type Persona } from '../login.ts';
import { scrubReported } from '../observe.ts';
import { hideCut } from '../ui/inspect.ts';
import { classify, type Attempt, type Cause } from '../verdict.ts';
import type { WorkflowResult } from '../execute.ts';
import { freshIdentity, type Identity, type Snapshot, type Workflow } from '../workflow.ts';

/** Say is what every piece of text goes through before it is reported. */
export type Say = (text: string) => string;

/** Characters nobody can see. One in the middle of a password hides it from a
 *  search for the password, and the ones that turn text around can make a line in
 *  a terminal read as something else. */
const UNSEEN = /[\u0000-\u0008\u000b-\u001f\u007f-\u009f\u00ad\u200b-\u200f\u2028-\u202e\u2060-\u206f\ufeff]/g;

/** sayer cleans a text and then takes out every secret the workflow could have
 *  typed: the people's credentials, the card and password this run makes up, and
 *  an answer the manifest gives for a field that asks for one. hideCut is the
 *  second line, for a text something else had already cut. The identities are read
 *  each time, because a retry makes up another one. */
export function sayer(
  workflow: Workflow, personas: readonly Persona[] = [],
  identities: readonly Identity[] = [freshIdentity(workflow.name)],
): Say {
  const known = [
    ...personas.flatMap((persona) => credentialsOf(persona)),
    ...Object.entries(workflow.answers ?? {})
      .filter(([field]) => /pass|secret|token|code|pin\b|card|cvc|cvv|key/i.test(field))
      .map(([, answer]) => answer),
  ];
  return (text) => {
    const secrets = [...known, ...identities.flatMap((made) => [made.password, made.card])];
    return hideCut(scrubReported(text.replace(UNSEEN, ''), secrets), secrets);
  };
}

/** judged reaches the verdict on what the screen really says and words it from
 *  what may be reported, because the sentences quote the screen and cut it short. */
export function judged<T extends { readonly cause: Cause; readonly detail: string }>(
  judge: (snapshot: Snapshot) => T, snapshot: Snapshot, say: Say,
): T {
  const real = judge(snapshot);
  const told = judge({ ...snapshot, text: say(snapshot.text) });
  return told.cause === real.cause ? told : real;
}

/** nativeResult is the one place the result of a phone or a desktop workflow is
 *  put together, so no text gets into a report by a way round the redaction. The
 *  length is cut here too, after it. */
export function nativeResult(raw: {
  readonly workflow: Workflow; readonly attempts: readonly Attempt[];
  readonly steps: readonly string[]; readonly started: number; readonly video?: string | undefined;
}, say: Say): WorkflowResult {
  return {
    workflow: raw.workflow.name,
    outcome: classify(raw.attempts.map((a) => ({ ...a, detail: clipReported(say(a.detail)) }))),
    steps: raw.steps.map(say),
    evidence: { console: [], failed: [], ...(raw.video ? { video: raw.video } : {}) },
    durationMs: Date.now() - raw.started,
    startedAt: new Date(raw.started).toISOString(),
    finishedAt: new Date().toISOString(),
  };
}
