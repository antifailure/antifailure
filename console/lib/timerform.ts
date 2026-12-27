// The form of the timer, when two people have it open.
//
// The form holds only what this person changed. Every other field shows what is
// saved, also after a reload. When something else is saved while there are changes
// in the form, the person is asked, and nothing is written over it before that.

import type { AlertSettings } from "./alertshapes.ts";

export interface TimerFields {
  time: string;
  timeZone: string;
  /** As typed, with commas between. */
  workflows: string;
  workflowFile: string;
}

/** What is saved, the way alerts.setTimer is told what this person saw. */
export type Saved = Omit<NonNullable<AlertSettings["timer"]>, "nextAt"> | null;

export interface Draft {
  mine: Partial<TimerFields>;
  /** What was saved when the first change was made, or when the person last chose. */
  seen: Saved;
}

export const untouched: Draft = { mine: {}, seen: null };

const isTouched = (draft: Draft): boolean => Object.keys(draft.mine).length > 0;

export function savedOf(timer: AlertSettings["timer"]): Saved {
  if (timer === null) return null;
  const { time, timeZone, workflows, workflowFile } = timer;
  return { time, timeZone, workflows, workflowFile };
}

/** What the fields show when nobody changed them. */
export function fieldsOf(saved: Saved, localZone: string): TimerFields {
  return saved === null
    ? { time: "02:30", timeZone: localZone, workflows: "", workflowFile: "antifailure.yml" }
    : { ...saved, workflows: saved.workflows.join(", ") };
}

export function typed(draft: Draft, saved: Saved, part: Partial<TimerFields>): Draft {
  return { mine: { ...draft.mine, ...part }, seen: isTouched(draft) ? draft.seen : saved };
}

const same = (a: Saved, b: Saved): boolean =>
  a === null || b === null
    ? a === b
    : a.time === b.time && a.timeZone === b.timeZone && a.workflowFile === b.workflowFile &&
      JSON.stringify(a.workflows) === JSON.stringify(b.workflows);

/** Whether something else was saved while there are changes in the form. */
export function changedMeanwhile(draft: Draft, saved: Saved): boolean {
  return isTouched(draft) && !same(draft.seen, saved);
}

/** Whether every change in the form is what is saved, so there is none. */
export function isSettled(draft: Draft, saved: Saved): boolean {
  if (saved === null) return false;
  const fields = fieldsOf(saved, saved.timeZone);
  return isTouched(draft) &&
    (Object.keys(draft.mine) as (keyof TimerFields)[]).every((key) => draft.mine[key] === fields[key]);
}

/** What the save says this person saw. */
export function seenBy(draft: Draft, saved: Saved): Saved {
  return isTouched(draft) ? draft.seen : saved;
}

/** The form after a save. `sent` is what it held when the person pressed Save, and
 *  what they typed since then stays. */
export function afterSave(draft: Draft, sent: TimerFields, saved: NonNullable<Saved>): Draft {
  const since = Object.entries(draft.mine).filter(([key, value]) => value !== sent[key as keyof TimerFields]);
  return { mine: { ...fieldsOf(saved, saved.timeZone), ...Object.fromEntries(since) }, seen: saved };
}

/** The saved timer in one sentence, for the person who has to choose. */
export function savedSentence(saved: Saved): string {
  if (saved === null) return "It is now off.";
  const which = saved.workflows.length === 0 ? "all workflows" : saved.workflows.join(", ");
  return `It now runs at ${saved.time}, ${saved.timeZone.replaceAll("_", " ")}, with ${which}, from ${saved.workflowFile}.`;
}
