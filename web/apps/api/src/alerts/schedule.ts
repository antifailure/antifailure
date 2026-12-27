// When a timer is due next.
//
// A timer is a time on a clock on a wall, such as 02:30 in Berlin, and a wall
// clock skips an hour once a year and repeats one. Each calendar day has exactly
// one instant here: a time that is skipped runs as much later as the clock
// jumped, and a time that comes twice runs the first time.

const HOUR_MS = 60 * 60 * 1000
const DAY_MS = 24 * HOUR_MS

/** One format for each time zone there is, by the name Intl gives it. Intl takes
 *  a name in any mix of letter cases, so a key somebody typed would let this grow
 *  without an end. Exported so that a test can count it. */
export const formats = new Map<string, Intl.DateTimeFormat>()

function formatFor(timeZone: string): Intl.DateTimeFormat {
  const known = formats.get(timeZone)
  if (known) return known
  const format = new Intl.DateTimeFormat('en-US', {
    timeZone, hourCycle: 'h23',
    year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: 'numeric', second: 'numeric',
  })
  formats.set(format.resolvedOptions().timeZone, format)
  return format
}

/** The one name of a time zone, such as Europe/Berlin for EUROPE/berlin, or null
 *  when there is no such zone. An offset such as +02:00 is not a zone, because it
 *  is wrong for half of the year. This is what is stored. */
export function canonicalTimeZone(name: string): string | null {
  if (!/^[A-Za-z][A-Za-z0-9_+/-]{0,63}$/.test(name)) return null
  try {
    return new Intl.DateTimeFormat('en-US', { timeZone: name }).resolvedOptions().timeZone
  } catch {
    return null
  }
}

/** What the wall clock shows at an instant, as if that were UTC. */
function wall(at: number, timeZone: string): number {
  const part: Record<string, number> = {}
  for (const { type, value } of formatFor(timeZone).formatToParts(at)) part[type] = Number(value)
  return Date.UTC(part.year!, part.month! - 1, part.day!, part.hour!, part.minute!, part.second!)
}

/** The instant a wall clock shows this. */
function instantOf(shown: number, timeZone: string): number {
  const before = wall(shown - DAY_MS, timeZone) - (shown - DAY_MS)
  const after = wall(shown + DAY_MS, timeZone) - (shown + DAY_MS)
  // The larger offset gives the earlier instant, which is the first of two.
  for (const offset of [Math.max(before, after), Math.min(before, after)]) {
    if (wall(shown - offset, timeZone) === shown) return shown - offset
  }
  return shown - before
}

/** The first time after `after` that the clock of `timeZone` shows `atMinute`. */
export function nextFireAt(atMinute: number, timeZone: string, after: Date): Date {
  const now = Math.floor(after.getTime() / 1000) * 1000
  const midnight = Math.floor(wall(now, timeZone) / DAY_MS) * DAY_MS
  for (let day = -1; day <= 3; day += 1) {
    const at = instantOf(midnight + day * DAY_MS + atMinute * 60_000, timeZone)
    if (at > after.getTime()) return new Date(at)
  }
  throw new Error(`no next time for ${atMinute} in ${timeZone}`)
}
