/** A zero character, or half of a character that takes two. */
const REFUSED = /[\0\p{Surrogate}]/u

/**
 * What a machine sent, with nothing in it that the database refuses.
 *
 * A zero character fits in no text column and in no document. Half of a
 * character that takes two, which is what is left of an emoji cut in the
 * middle, fits in no document. JSON carries both, and they arrive for ordinary
 * reasons: an engine reports what a customer's own containers and pages say.
 *
 * Each becomes the sign for a character that could not be shown, and everything
 * else stays as it was sent: a value that holds none is answered as the very
 * same value. A person at a form can be told to take it out and send it again.
 * An engine sends the same batch again, forever.
 */
export function storable<T>(value: T): T {
  return holdsOne(value) ? (replaced(value) as T) : value
}

/** A loop with a list and not a function calling itself, because every value
 *  comes through here and how deep one goes is the sender's choice. */
function holdsOne(value: unknown): boolean {
  const left: unknown[] = [value]
  while (left.length > 0) {
    const v = left.pop()
    if (typeof v === 'string') {
      if (REFUSED.test(v)) return true
    } else if (v !== null && typeof v === 'object') {
      for (const [key, inside] of Object.entries(v)) left.push(key, inside)
    }
  }
  return false
}

function replaced(value: unknown): unknown {
  if (typeof value === 'string') return value.replace(new RegExp(REFUSED, 'gu'), '\ufffd')
  if (Array.isArray(value)) return value.map((inside) => replaced(inside))
  if (value !== null && typeof value === 'object') {
    return Object.fromEntries(Object.entries(value).map(([key, inside]) => [replaced(key), replaced(inside)]))
  }
  return value
}
