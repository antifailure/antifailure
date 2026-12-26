/**
 * Which recording a link opens, and at which second.
 *
 * /runs?run=<run>&file=<artifact>&at=<second>. All of it is in the query,
 * because the way through the sign in keeps a path and a query and drops
 * whatever follows a #, which is where a browser would look for a time.
 */
export interface Moment {
  file: string;
  /** Null when the link names no second, or one that is not a second. An older
   *  af knows none, and then the video opens at its start and claims nothing. */
  at: number | null;
}

/** A step is noted once it has been done, so the video starts before it. */
export const LEAD_SECONDS = 3;

const ID = /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i;

export function momentOf(params: { get(name: string): string | null }): Moment | null {
  const file = params.get("file");
  if (file === null || !ID.test(file)) return null;
  const at = params.get("at");
  return { file, at: at !== null && /^\d{1,5}(?:\.\d{1,3})?$/.test(at) ? Number(at) : null };
}

/** Where the video starts playing. A second past the end is not trusted
 *  further than the end. */
export function startOf(at: number | null, duration: number): number {
  if (at === null) return 0;
  const last = Number.isFinite(duration) ? Math.max(0, duration - 1) : Infinity;
  return Math.min(Math.max(0, at - LEAD_SECONDS), last);
}

/** What the player says about where it is. A step in the first seconds has no
 *  room before it, and the video then opens at its start. */
export function noteOf(workflow: string, at: number | null): string {
  if (at === null) return workflow;
  const lead = at >= LEAD_SECONDS ? ` The video starts ${LEAD_SECONDS} seconds before it.` : "";
  return `${workflow}. The last step happened at ${clock(at)}.${lead}`;
}

export function clock(seconds: number): string {
  const whole = Math.floor(seconds);
  return `${Math.floor(whole / 60)}:${String(whole % 60).padStart(2, "0")}`;
}
